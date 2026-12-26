package driverxml

import (
	"reflect"
	"testing"
)

func TestNetworkConnections(t *testing.T) {
	got, err := NetworkConnections([]byte(`<devicedata>
  <connections>
    <connection>
      <id>6001</id><connectionname>Device Control</connectionname><type>4</type>
      <classes>
        <class><classname>TCP</classname><ports>
          <port><number>23</number><auto_connect>True</auto_connect></port>
          <port><number>nope</number></port>
        </ports></class>
        <class><classname>udp</classname><ports><port><number>9131</number></port></ports></class>
      </classes>
    </connection>
    <connection><id>5001</id><connectionname>TV</connectionname><type>2</type></connection>
    <connection><id>x</id><type>4</type></connection>
    <connection><id>6002</id><connectionname>Discovery</connectionname><type> 4 </type></connection>
  </connections>
</devicedata>`))
	if err != nil {
		t.Fatal(err)
	}
	want := []NetworkConnection{
		{Binding: 6001, Name: "Device Control", Ports: []NetworkPort{
			{Number: 23, Type: "TCP", AutoConnect: true},
			{Number: 9131, Type: "UDP"},
		}},
		{Binding: 6002, Name: "Discovery"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("NetworkConnections = %+v, want %+v", got, want)
	}
}

func TestNetworkConnectionsNone(t *testing.T) {
	got, err := NetworkConnections([]byte(`<devicedata><name>x</name></devicedata>`))
	if err != nil || got != nil {
		t.Errorf("NetworkConnections = %+v, %v; want none", got, err)
	}
}
